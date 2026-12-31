package splitllm

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrRevoked reports that the worker observed a revocation broadcast or a
	// disabled/stale shared state before sending or adopting a result.
	ErrRevoked = errors.New("splitllm: external execution revoked")
	// ErrStale reports a generation, digest, policy revision or binding
	// snapshot mismatch. Results from stale calls are never adopted.
	ErrStale = errors.New("splitllm: external binding snapshot is stale")
	// ErrDeadline reports an expired layer deadline before send or write-back.
	ErrDeadline = errors.New("splitllm: external layer deadline expired")
	// ErrCapacity reports that the deployment concurrency limit is reached.
	ErrCapacity = errors.New("splitllm: external concurrency limit reached")
	// ErrRateLimit reports that the deployment request-rate limit is reached.
	ErrRateLimit = errors.New("splitllm: external request rate limit reached")
	// ErrCostLimit reports that a provider result exceeds the per-call cost cap.
	ErrCostLimit = errors.New("splitllm: external cost limit exceeded")
	// ErrSecretUnavailable reports a missing server-side credential; no send.
	ErrSecretUnavailable = errors.New("splitllm: external credential is unavailable")
	// ErrWorkerIncomplete reports a skeleton without a source, invoker or writer.
	ErrWorkerIncomplete = errors.New("splitllm: external worker is incomplete")
	// ErrSendDenied reports the pre-send guard rejected the call.
	ErrSendDenied = errors.New("splitllm: external send denied")
	// ErrWriteBackDenied reports the pre-write-back guard rejected the result.
	ErrWriteBackDenied = errors.New("splitllm: external write-back denied")
	// ErrCallAlreadyClaimed reports that the persisted attempt was already
	// moved to running (or is otherwise no longer sendable) so a redelivered
	// outbox job must not invoke the provider a second time.
	ErrCallAlreadyClaimed = errors.New("splitllm: external call is already claimed")
	// ErrCallNotActive reports that the attempt is cancelled, superseded,
	// already terminal or no longer part of a generating batch. No send occurs.
	ErrCallNotActive = errors.New("splitllm: external call is not active")
	// ErrInvocationFailed is the fixed safe error returned when the provider
	// invoker fails without a recognized safe classification. Raw provider or
	// transport error text is never echoed to callers, logs or persisted
	// tracking.
	ErrInvocationFailed = errors.New("splitllm: external invocation failed")
	// ErrPricingUnavailable reports that the selected profile has no positive
	// token pricing. No send occurs: unknown cost is never treated as zero.
	ErrPricingUnavailable = errors.New("splitllm: external pricing is unavailable")
	// ErrBudgetExceeded reports that the pre-call worst-case cost would exceed
	// the per-call cap or the per-tenant budget window. No send occurs.
	ErrBudgetExceeded = errors.New("splitllm: external budget exceeded")
	// ErrCostUnknown reports that a provider response did not carry usable
	// usage for a billable call. The result is not adopted.
	ErrCostUnknown = errors.New("splitllm: external cost is unknown")
)

// Job is the outbox payload handed to the in-process worker. It carries only
// identifiers, binding snapshots and non-secret metadata; credentials and
// template bodies are resolved on the server at send time.
type Job struct {
	ID             string
	TenantID       string
	WorkspaceID    string
	ProjectID      string
	BatchID        string
	AttemptID      string
	CallID         string
	SourceKind     string
	SourceID       string
	SourceRev      int64
	BaselineID     string
	SnapshotHash   string
	Step           string
	Attempt        int
	Executor       string
	ProfileID      string
	AgentID        string
	Generation     int64
	PolicyRev      int64
	Model          string
	TemplateDigest string
	ActorID        string
	Deadline       time.Time
	// QueuedAt is when the job was enqueued. The worker uses it to measure
	// queue wait latency; it is not part of the binding snapshot.
	QueuedAt time.Time
	// AttemptRev is the optimistic revision of the attempt row the worker is
	// allowed to send (checked under the scope lock before pending->running)
	// and later to write back (checked by the conditional update). BeginCall
	// advances it to the running revision.
	AttemptRev int64
	// QueueTries is the outbox lease counter captured at claim time and used
	// by Ack to fence completion/failure against the current lease.
	QueueTries int
	// Input is the restricted split layer input JSON (collabv1.SplitLayerInput:
	// schema, step, source, parents, constraints and remaining quota, plus the
	// server-owned batch id and optional existing primary id). The worker
	// carries it opaquely; the adapter decodes, desensitizes and validates it
	// before any egress and never sends batch ids, existing primary ids or
	// other real identifiers.
	Input json.RawMessage
}

// Validate checks the minimum fields needed before any pre-send check.
func (j Job) Validate() error {
	if j.TenantID == "" || j.WorkspaceID == "" || j.BatchID == "" || j.CallID == "" || j.AttemptID == "" {
		return fmt.Errorf("splitllm: job identity is incomplete")
	}
	if j.Executor != "" && j.Executor != "external" {
		return fmt.Errorf("splitllm: job executor must be external")
	}
	if j.Step == "" || j.ProfileID == "" || j.AgentID == "" || j.Generation < 1 || j.PolicyRev < 1 {
		return fmt.Errorf("splitllm: job binding snapshot is incomplete")
	}
	if j.Model == "" || j.TemplateDigest == "" {
		return fmt.Errorf("splitllm: job model snapshot is incomplete")
	}
	if j.ActorID == "" {
		return fmt.Errorf("splitllm: job initiator is missing")
	}
	return nil
}

// Invocation is the server-side call material passed in memory to the
// provider invoker. Secret is resolved from SecretRef immediately before use
// and must never be serialized, logged or stored in queue/daemon payloads.
type Invocation struct {
	Job                          Job
	BaseURL                      string
	Secret                       string
	Model                        string
	TemplateID                   string
	TemplateVersion              int64
	TemplateBody                 string
	TemplateDigest               string
	MaxInputBytes                int64
	MaxOutputTokens              int
	MaxCostPerCallMicros         int64
	InputMicrosPerMillionTokens  int64
	OutputMicrosPerMillionTokens int64
	// OnRequestWritten, when non-nil, is invoked once the HTTP request bytes
	// have been written to the provider connection. Tenant-mode sends use it
	// to release the shared tenant fence before waiting for the response.
	OnRequestWritten func()
}

// Result is the invoker's provider outcome. It carries only metadata and the
// validated output; raw provider bodies, messages, headers and exceptions are
// never included.
type Result struct {
	ProviderStatus int
	Output         []byte
	ErrorCode      string
	Retryable      bool
	CostMicros     int64
	// RetryAfter is the provider-requested minimum delay before a retry.
	RetryAfter time.Duration
	// StatusClass is the coarse provider status class (2xx, 429, 4xx, 5xx or
	// none for pre-response failures). It carries no body or header content.
	StatusClass string
	// DurationMS is the provider call duration in milliseconds.
	DurationMS int64
	// InputTokens and OutputTokens are the provider-reported token usage.
	InputTokens  int64
	OutputTokens int64
	// UsageKnown reports whether the provider returned usable usage. A
	// billable success without known usage is never adopted.
	UsageKnown bool
	// InputDigest is a tenant-keyed digest of the desensitized prompt payload.
	InputDigest string
	// ResultDigest is a tenant-keyed digest of the canonical validated output.
	ResultDigest string
}

// Invoker performs exactly one external inference call. Nil invoker keeps the
// worker fail-closed with zero egress.
type Invoker interface {
	Invoke(ctx context.Context, call Invocation) (Result, error)
}

// JobSource claims the next queued external outbox job. Returning (nil, nil)
// means the queue is idle.
type JobSource interface {
	Claim(ctx context.Context) (*Job, error)
}

// Writer persists the adopted result inside the caller-owned transaction that
// must re-check the current generation and call id. Nil keeps results dropped.
type Writer interface {
	WriteBack(ctx context.Context, job Job, result Result) error
}

// CallLocker atomically claims one persisted attempt under its scope lock
// before the provider call: it verifies attempt id, optimistic revision and
// deadline, moves pending to running persisting the call id, then releases the
// lock before returning. An error prevents the invocation (duplicate delivery,
// stale revision, cancelled or expired attempt).
type CallLocker interface {
	BeginCall(ctx context.Context, job *Job) error
}

// Acker finalizes the claimed outbox row after Process returns. Returning an
// error is ignored so lease expiry remains the recovery path.
type Acker interface {
	Ack(ctx context.Context, job Job, processErr error) error
}

// Guard revalidates identity, permissions, tenant/project, policy revision,
// binding and snapshot before send and before write-back.
type Guard struct {
	AuthorizeSend      func(ctx context.Context, job Job) error
	AuthorizeWriteBack func(ctx context.Context, job Job) error
}

// TenantScope is the immutable per-tenant configuration, state and workspace
// policy revision resolved for one job in tenant mode.
type TenantScope struct {
	Config    Config
	State     SharedState
	PolicyRev int64
}

// TenantScopeState is the lightweight current state used to detect that an
// in-flight call's tenant or workspace scope changed.
type TenantScopeState struct {
	Enabled    bool
	Generation int64
	PolicyRev  int64
}

// TenantLease is the effective scope resolved under a shared tenant fence plus
// the release callback. For a send lease Release must run once the request
// bytes have been written (or the send aborted); for a write-back lease it
// must run after the write-back commits.
type TenantLease struct {
	Scope   TenantScope
	Release func()
}

// TenantGate is the tenant-mode boundary between the split worker and the
// per-tenant resolver. Every method reads the primary database and fails
// closed; sends and write-backs run under the shared tenant read fence that
// conflicts with tenant configuration writes.
type TenantGate interface {
	// ResolveForJob resolves the immutable tenant scope for the job after
	// verifying the job's tenant/workspace ownership.
	ResolveForJob(ctx context.Context, job Job) (TenantScope, error)
	// LockSend acquires the shared tenant fence, re-resolves and revalidates
	// the job under it, and returns the effective scope plus release.
	LockSend(ctx context.Context, job Job) (TenantLease, error)
	// LockWriteBack acquires the shared tenant fence for the write-back and
	// revalidates the job; Release runs after the write-back commits.
	LockWriteBack(ctx context.Context, job Job) (TenantLease, error)
	// CheckScope returns the current generation, policy revision and enabled
	// flag for a tenant/workspace so the worker can cancel in-flight calls.
	CheckScope(ctx context.Context, tenantID, workspaceID string) (TenantScopeState, error)
	// MarkGenerationUnavailable persists a provider authentication or
	// configuration failure for the job's tenant and generation. Every
	// instance and restart fails closed for that generation until an explicit
	// configuration change advances it.
	MarkGenerationUnavailable(ctx context.Context, job Job) error
}

// WorkerOptions configures the in-process external split worker skeleton.
type WorkerOptions struct {
	LocalConfig  func() (Config, error)
	State        StateStore
	Secrets      SecretResolver
	Guard        Guard
	Invoker      Invoker
	Writer       Writer
	Source       JobSource
	Locker       CallLocker
	Acker        Acker
	Now          func() time.Time
	PollInterval time.Duration
	Clock        func() time.Time
	// TenantGate, when non-nil, selects tenant mode: every job resolves its own
	// tenant Config/SharedState from the primary database and sends and
	// write-backs run under the shared tenant fence. LocalConfig and State are
	// ignored in tenant mode.
	TenantGate TenantGate
}

type activeCall struct {
	cancel      context.CancelFunc
	done        chan struct{}
	once        sync.Once
	tenantID    string
	workspaceID string
	generation  int64
	policyRev   int64
	release     func()
	// tenant is the normalized per-tenant accounting key; reserved is the
	// pre-call worst-case cost reservation held for that tenant.
	tenant   string
	reserved int64
}

func (c *activeCall) cancelNow() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		if c.done != nil {
			close(c.done)
		}
		if c.cancel != nil {
			c.cancel()
		}
	})
}

type pinnedSecret struct {
	ref         string
	fingerprint string
}

// Worker is the in-process skeleton that claims external split jobs, checks
// the local/shared configuration, cancels in-flight calls on revocation or
// generation switch and rechecks before write-back. It performs no network
// egress by itself: only an explicitly injected Invoker is called.
type Worker struct {
	localConfig  func() (Config, error)
	state        StateStore
	tenantGate   TenantGate
	secrets      SecretResolver
	guard        Guard
	invoker      Invoker
	writer       Writer
	source       JobSource
	locker       CallLocker
	acker        Acker
	now          func() time.Time
	pollInterval time.Duration

	refreshMu sync.Mutex
	mu        sync.Mutex
	active    map[string]*activeCall
	revokedCh chan struct{}
	revoked   bool
	sendTimes []time.Time
	// Per-tenant isolation state. A tenant cannot consume more than its own
	// concurrency, request-rate or spend budget even when the deployment has
	// spare capacity.
	activeByTenant    map[string]int
	sendTimesByTenant map[string][]time.Time
	tenantSpend       map[string][]costEntry
	tenantReserved    map[string]int64
	costWindow        time.Duration
	metrics           workerMetrics

	pinnedSecrets      map[string]pinnedSecret
	revokedScopes      map[string]bool
	revokedGenerations map[string]bool
}

// NewWorker builds the worker from the given options.
func NewWorker(opts WorkerOptions) *Worker {
	now := opts.Now
	if now == nil {
		now = opts.Clock
	}
	if now == nil {
		now = time.Now
	}
	interval := opts.PollInterval
	if interval <= 0 {
		interval = time.Second
	}
	return &Worker{
		localConfig:        opts.LocalConfig,
		state:              opts.State,
		tenantGate:         opts.TenantGate,
		secrets:            opts.Secrets,
		guard:              opts.Guard,
		invoker:            opts.Invoker,
		writer:             opts.Writer,
		source:             opts.Source,
		locker:             opts.Locker,
		acker:              opts.Acker,
		now:                now,
		pollInterval:       interval,
		active:             map[string]*activeCall{},
		revokedCh:          make(chan struct{}),
		activeByTenant:     map[string]int{},
		sendTimesByTenant:  map[string][]time.Time{},
		tenantSpend:        map[string][]costEntry{},
		tenantReserved:     map[string]int64{},
		pinnedSecrets:      map[string]pinnedSecret{},
		revokedScopes:      map[string]bool{},
		revokedGenerations: map[string]bool{},
	}
}

// Complete reports whether source, invoker and writer are all wired.
func (w *Worker) Complete() bool {
	return w != nil && w.source != nil && w.invoker != nil && w.writer != nil
}

// BroadcastRevocation immediately cancels every in-flight call and prevents
// new sends until a later successful RefreshState observes a matching active
// configuration. A generation switch or disable observed by RefreshState uses
// the same path.
func (w *Worker) BroadcastRevocation() {
	if w == nil {
		return
	}
	w.refreshMu.Lock()
	defer w.refreshMu.Unlock()
	w.mu.Lock()
	w.revokeLocked()
	w.mu.Unlock()
}

func (w *Worker) revokeLocked() {
	w.revoked = true
	close(w.revokedCh)
	w.revokedCh = make(chan struct{})
	for _, call := range w.active {
		call.cancelNow()
	}
}

// ActiveCalls reports the number of in-flight external calls.
func (w *Worker) ActiveCalls() int {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.active)
}

// RefreshState reloads the local configuration and the shared PG state. Any
// disabled flag, generation mismatch, local digest mismatch, missing permit or
// validation failure revokes all in-flight calls and keeps new sends blocked.
// In tenant mode it re-checks the current scope of every in-flight call from
// the primary database and cancels only calls whose own tenant, workspace,
// generation or policy revision changed; other tenants and workspaces stay
// unaffected.
func (w *Worker) RefreshState(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if w.tenantGate != nil {
		w.refreshTenantScopes(ctx)
		return nil
	}
	if w.state == nil || w.localConfig == nil {
		w.BroadcastRevocation()
		return ErrRevoked
	}
	w.refreshMu.Lock()
	defer w.refreshMu.Unlock()
	cfg, err := w.loadActiveConfig()
	if err != nil {
		w.revokeCurrent()
		return err
	}
	if _, err := w.resolveVerifiedSecret(ctx, "", cfg); err != nil {
		w.revokeCurrent()
		return err
	}
	state, err := w.state.Load(ctx)
	if err != nil {
		w.revokeCurrent()
		return ErrRevoked
	}
	if err := state.validate(); err != nil {
		w.revokeCurrent()
		return ErrRevoked
	}
	if !state.Enabled || state.Generation != cfg.Generation || state.Generation < 1 || state.Digest != cfg.Digest() {
		w.revokeCurrent()
		return ErrRevoked
	}
	w.mu.Lock()
	w.revoked = false
	w.mu.Unlock()
	return nil
}

// revokeCurrent marks the worker revoked while the caller holds refreshMu.
func (w *Worker) revokeCurrent() {
	w.mu.Lock()
	w.revokeLocked()
	w.mu.Unlock()
}

// refreshTenantScopes cancels only the in-flight calls whose tenant/workspace
// scope is disabled or whose generation or policy revision moved on.
func (w *Worker) refreshTenantScopes(ctx context.Context) {
	w.mu.Lock()
	calls := make([]*activeCall, 0, len(w.active))
	for _, call := range w.active {
		if call != nil && call.tenantID != "" {
			calls = append(calls, call)
		}
	}
	w.mu.Unlock()
	if len(calls) == 0 {
		return
	}
	type scopeKey struct{ tenantID, workspaceID string }
	states := map[scopeKey]TenantScopeState{}
	failed := map[scopeKey]bool{}
	for _, call := range calls {
		key := scopeKey{call.tenantID, call.workspaceID}
		state, ok := states[key]
		if !failed[key] && !ok {
			resolved, err := w.tenantGate.CheckScope(ctx, call.tenantID, call.workspaceID)
			if err != nil {
				failed[key] = true
			} else {
				states[key] = resolved
				state = resolved
				ok = true
			}
		}
		if failed[key] || !ok {
			// A transient primary read failure cancels the affected in-flight
			// calls fail-closed but does not permanently revoke the scope;
			// the next send revalidates from primary rows under the fence.
			call.cancelNow()
			continue
		}
		invalid := !state.Enabled || state.Generation != call.generation || state.PolicyRev != call.policyRev
		if !invalid {
			continue
		}
		w.mu.Lock()
		w.revokedScopes[tenantScopeKey(call.tenantID, call.workspaceID, call.generation, call.policyRev)] = true
		w.mu.Unlock()
		call.cancelNow()
	}
	if len(states) > 0 {
		w.mu.Lock()
		for key, state := range states {
			prefix := key.tenantID + "|" + key.workspaceID + "|"
			for revoked := range w.revokedScopes {
				if !strings.HasPrefix(revoked, prefix) {
					continue
				}
				var gen, policy int64
				if _, err := fmt.Sscanf(strings.TrimPrefix(revoked, prefix), "%d|%d", &gen, &policy); err != nil {
					continue
				}
				if gen < state.Generation || (gen == state.Generation && policy < state.PolicyRev) {
					delete(w.revokedScopes, revoked)
				}
			}
			genPrefix := key.tenantID + "|"
			for revoked := range w.revokedGenerations {
				if !strings.HasPrefix(revoked, genPrefix) {
					continue
				}
				var gen int64
				if _, err := fmt.Sscanf(strings.TrimPrefix(revoked, genPrefix), "%d", &gen); err != nil {
					continue
				}
				if gen < state.Generation {
					delete(w.revokedGenerations, revoked)
				}
			}
		}
		w.mu.Unlock()
	}
}

func (w *Worker) loadActiveConfig() (Config, error) {
	if w == nil || w.localConfig == nil {
		return Config{}, ErrRevoked
	}
	cfg, err := w.localConfig()
	if err != nil {
		return Config{}, ErrRevoked
	}
	cfg = cfg.clone()
	cfg.Normalize()
	if err := cfg.Validate(); err != nil || !cfg.Enabled {
		return Config{}, ErrRevoked
	}
	return cfg, nil
}

// checkSharedState verifies the shared row still matches the local config and
// the job's generation/policy snapshot.
func (w *Worker) checkSharedState(ctx context.Context, cfg Config, job Job) (SharedState, error) {
	if w.state == nil {
		return SharedState{}, ErrRevoked
	}
	state, err := w.state.Load(ctx)
	if err != nil {
		return SharedState{}, ErrRevoked
	}
	if err := state.validate(); err != nil {
		return SharedState{}, ErrRevoked
	}
	if !state.Enabled || state.Generation != cfg.Generation || state.Digest != cfg.Digest() {
		return SharedState{}, ErrRevoked
	}
	if job.Generation != cfg.Generation || job.PolicyRev != state.Rev {
		return SharedState{}, ErrStale
	}
	return state, nil
}

func (w *Worker) isRevoked() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.revoked
}

// resolveVerifiedSecret resolves the credential server-side and verifies that
// it matches the credential version bound to this generation. A same-reference
// credential rotation without a generation bump, or a mismatch between
// instances sharing one generation, is rejected without exposing the value.
// Fingerprints are isolated per tenant/generation in tenant mode.
func (w *Worker) resolveVerifiedSecret(ctx context.Context, scopeKey string, cfg Config) (string, error) {
	if w == nil || w.secrets == nil {
		return "", ErrSecretUnavailable
	}
	secret, err := w.secrets.ResolveSecret(ctx, cfg.SecretRef)
	if err != nil || strings.TrimSpace(secret) == "" {
		return "", ErrSecretUnavailable
	}
	fingerprint := SecretFingerprint(secret)
	if bound := cfg.SecretFingerprint(); bound != "" {
		if subtle.ConstantTimeCompare([]byte(bound), []byte(fingerprint)) != 1 {
			return "", ErrStale
		}
		return secret, nil
	}
	key := scopeKey + "|" + cfg.SecretRef + "|" + strconv.FormatInt(cfg.Generation, 10)
	w.mu.Lock()
	defer w.mu.Unlock()
	pinned, ok := w.pinnedSecrets[key]
	if !ok {
		w.pinnedSecrets[key] = pinnedSecret{ref: cfg.SecretRef, fingerprint: fingerprint}
		return secret, nil
	}
	if subtle.ConstantTimeCompare([]byte(pinned.fingerprint), []byte(fingerprint)) != 1 {
		return "", ErrStale
	}
	return secret, nil
}

type callScope struct {
	cfg        Config
	state      SharedState
	policyRev  int64
	tenantMode bool
}

func tenantScopeKey(tenantID, workspaceID string, generation, policyRev int64) string {
	return tenantID + "|" + workspaceID + "|" + strconv.FormatInt(generation, 10) + "|" + strconv.FormatInt(policyRev, 10)
}

func checkTenantScope(scope TenantScope, job Job) error {
	if !scope.State.Enabled || !scope.Config.Enabled || !scope.Config.Allows(job.TenantID, job.WorkspaceID) {
		return ErrRevoked
	}
	if scope.State.Generation != job.Generation || scope.Config.Generation != job.Generation {
		return ErrStale
	}
	if scope.PolicyRev < 1 || scope.PolicyRev != job.PolicyRev {
		return ErrStale
	}
	cfg := scope.Config.clone()
	cfg.Normalize()
	if scope.State.Digest != "" && scope.State.Digest != cfg.Digest() {
		return ErrStale
	}
	return nil
}

func tenantGenerationKey(tenantID string, generation int64) string {
	return tenantID + "|" + strconv.FormatInt(generation, 10)
}

func (w *Worker) isScopeRevokedLocked(job Job) bool {
	if w.tenantGate == nil {
		return w.revoked
	}
	if w.revoked {
		return true
	}
	if w.revokedGenerations[tenantGenerationKey(job.TenantID, job.Generation)] {
		return true
	}
	return w.revokedScopes[tenantScopeKey(job.TenantID, job.WorkspaceID, job.Generation, job.PolicyRev)]
}

func (w *Worker) isScopeRevoked(job Job) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.isScopeRevokedLocked(job)
}

func (w *Worker) activeForScopeLocked(tenantID string, tenantMode bool) int {
	if !tenantMode {
		return len(w.active)
	}
	count := 0
	for _, call := range w.active {
		if call != nil && call.tenantID == tenantID {
			count++
		}
	}
	return count
}

func (w *Worker) rateKey(job Job, tenantMode bool) string {
	if tenantMode {
		return job.TenantID
	}
	return ""
}

// resolveInvocation validates the job against the active configuration and
// resolves server-side credentials. It never returns credential material in an
// error.
func (w *Worker) resolveInvocation(ctx context.Context, job Job) (Invocation, *activeCall, <-chan struct{}, callScope, error) {
	if err := job.Validate(); err != nil {
		return Invocation{}, nil, nil, callScope{}, fmt.Errorf("%w: %v", ErrSendDenied, err)
	}
	if w.tenantGate != nil {
		return w.resolveTenantInvocation(ctx, job)
	}
	cfg, err := w.loadActiveConfig()
	if err != nil {
		return Invocation{}, nil, nil, callScope{}, err
	}
	if !cfg.Allows(job.TenantID, job.WorkspaceID) {
		return Invocation{}, nil, nil, callScope{}, ErrRevoked
	}
	state, err := w.checkSharedState(ctx, cfg, job)
	if err != nil {
		return Invocation{}, nil, nil, callScope{}, err
	}
	profile, tpl, ok := cfg.Profile(job.ProfileID)
	if !ok || !ProfileSupportsStep(profile, job.Step) || profile.Model != job.Model ||
		profile.TemplateDigest != job.TemplateDigest || tpl.ID != profile.TemplateID || tpl.Version != profile.TemplateVersion {
		return Invocation{}, nil, nil, callScope{}, ErrStale
	}
	if profile.MaxCostPerCallMicros > 0 && profile.MaxCostPerCallMicros > cfg.Limits.MaxCostPerCallMicros {
		return Invocation{}, nil, nil, callScope{}, ErrStale
	}
	if !job.Deadline.IsZero() && !w.now().Before(job.Deadline) {
		return Invocation{}, nil, nil, callScope{}, ErrDeadline
	}
	if w.guard.AuthorizeSend != nil {
		if err := w.guard.AuthorizeSend(ctx, job); err != nil {
			return Invocation{}, nil, nil, callScope{}, fmt.Errorf("%w: %v", ErrSendDenied, err)
		}
	}
	if w.secrets == nil {
		return Invocation{}, nil, nil, callScope{}, ErrSecretUnavailable
	}
	secret, err := w.resolveVerifiedSecret(ctx, "", cfg)
	if err != nil {
		return Invocation{}, nil, nil, callScope{}, err
	}
	return w.registerInvocation(job, cfg, state, state.Rev, secret, profile, tpl, nil)
}

// resolveTenantInvocation resolves the immutable tenant scope from the primary
// database, takes the shared tenant send fence, revalidates under it and
// registers the in-flight call. The fence is released once the request bytes
// have been written (via Invocation.OnRequestWritten) or on abort.
func (w *Worker) resolveTenantInvocation(ctx context.Context, job Job) (Invocation, *activeCall, <-chan struct{}, callScope, error) {
	pre, err := w.tenantGate.ResolveForJob(ctx, job)
	if err != nil {
		return Invocation{}, nil, nil, callScope{}, err
	}
	if err := checkTenantScope(pre, job); err != nil {
		return Invocation{}, nil, nil, callScope{}, err
	}
	if w.isScopeRevoked(job) {
		return Invocation{}, nil, nil, callScope{}, ErrRevoked
	}
	lease, err := w.tenantGate.LockSend(ctx, job)
	if err != nil {
		return Invocation{}, nil, nil, callScope{}, err
	}
	release := onceRelease(lease.Release)
	scope := lease.Scope
	if err := checkTenantScope(scope, job); err != nil {
		release()
		return Invocation{}, nil, nil, callScope{}, err
	}
	cfg := scope.Config.clone()
	cfg.Normalize()
	profile, tpl, ok := cfg.Profile(job.ProfileID)
	if !ok || !ProfileSupportsStep(profile, job.Step) || profile.Model != job.Model ||
		profile.TemplateDigest != job.TemplateDigest || tpl.ID != profile.TemplateID || tpl.Version != profile.TemplateVersion {
		release()
		return Invocation{}, nil, nil, callScope{}, ErrStale
	}
	if profile.MaxCostPerCallMicros > 0 && profile.MaxCostPerCallMicros > cfg.Limits.MaxCostPerCallMicros {
		release()
		return Invocation{}, nil, nil, callScope{}, ErrStale
	}
	if !job.Deadline.IsZero() && !w.now().Before(job.Deadline) {
		release()
		return Invocation{}, nil, nil, callScope{}, ErrDeadline
	}
	if w.guard.AuthorizeSend != nil {
		if err := w.guard.AuthorizeSend(ctx, job); err != nil {
			release()
			return Invocation{}, nil, nil, callScope{}, fmt.Errorf("%w: %v", ErrSendDenied, err)
		}
	}
	if w.secrets == nil {
		release()
		return Invocation{}, nil, nil, callScope{}, ErrSecretUnavailable
	}
	secret, err := w.resolveVerifiedSecret(ctx, job.TenantID, cfg)
	if err != nil {
		release()
		return Invocation{}, nil, nil, callScope{}, err
	}
	return w.registerInvocation(job, cfg, scope.State, scope.PolicyRev, secret, profile, tpl, release)
}

func onceRelease(release func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			if release != nil {
				release()
			}
		})
	}
}

// registerInvocation applies the pre-send concurrency, rate, budget, pricing
// and revocation guards for both legacy and tenant modes, records the
// in-flight call and returns the resolved invocation. The tenant fence
// release callback (when non-nil) is invoked on every rejection path.
func (w *Worker) registerInvocation(job Job, cfg Config, state SharedState, policyRev int64, secret string, profile Profile, tpl Template, release func()) (Invocation, *activeCall, <-chan struct{}, callScope, error) {
	tenantMode := w.tenantGate != nil
	reject := func(err error) (Invocation, *activeCall, <-chan struct{}, callScope, error) {
		if release != nil {
			release()
		}
		return Invocation{}, nil, nil, callScope{}, err
	}
	maxCostPerCall := cfg.Limits.MaxCostPerCallMicros
	if profile.MaxCostPerCallMicros > 0 && profile.MaxCostPerCallMicros < maxCostPerCall {
		maxCostPerCall = profile.MaxCostPerCallMicros
	}
	if profile.InputMicrosPerMillionTokens <= 0 || profile.OutputMicrosPerMillionTokens <= 0 {
		return reject(ErrPricingUnavailable)
	}
	worstCaseCost, costErr := WorstCaseCallCostMicros(
		worstCaseRequestBytes(tpl.Body, job.Input),
		profile.MaxOutputTokens,
		profile.InputMicrosPerMillionTokens,
		profile.OutputMicrosPerMillionTokens,
	)
	if costErr != nil {
		return reject(ErrPricingUnavailable)
	}
	tenant := tenantKey(job.TenantID)
	window := time.Duration(cfg.Limits.CostWindowMinutes) * time.Minute
	w.mu.Lock()
	if w.isScopeRevokedLocked(job) {
		w.mu.Unlock()
		return reject(ErrRevoked)
	}
	if tenantMode {
		// Tenant mode resolves one tenant's own configuration; concurrency is
		// bounded per tenant scope rather than across unrelated tenants.
		if w.activeForScopeLocked(job.TenantID, true) >= cfg.Limits.MaxConcurrency {
			w.mu.Unlock()
			return reject(ErrCapacity)
		}
	} else if len(w.active) >= cfg.Limits.MaxConcurrency {
		w.mu.Unlock()
		return reject(ErrCapacity)
	}
	if w.activeByTenant[tenant] >= cfg.Limits.MaxConcurrencyPerTenant {
		w.mu.Unlock()
		return reject(ErrCapacity)
	}
	now := w.now()
	if maxCostPerCall > 0 && worstCaseCost > maxCostPerCall {
		w.metrics.budgetRejections++
		w.metricTenantLocked(tenant).BudgetDenied++
		w.mu.Unlock()
		return reject(ErrBudgetExceeded)
	}
	spent := w.tenantSpendWithinWindowLocked(tenant, now, window)
	reserved := w.tenantReserved[tenant]
	budget := cfg.Limits.MaxCostPerTenantMicros
	if spent > budget || reserved > budget-spent || worstCaseCost > budget-spent-reserved {
		w.metrics.budgetRejections++
		w.metricTenantLocked(tenant).BudgetDenied++
		w.mu.Unlock()
		return reject(ErrBudgetExceeded)
	}
	cutoff := now.Add(-time.Minute)
	if !tenantMode {
		kept := w.sendTimes[:0]
		for _, t := range w.sendTimes {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		w.sendTimes = kept
		if len(w.sendTimes) >= cfg.Limits.MaxRequestsPerMinute {
			w.mu.Unlock()
			return reject(ErrRateLimit)
		}
	}
	limitPerMinute := cfg.Limits.MaxRequestsPerMinutePerTenant
	if tenantMode && cfg.Limits.MaxRequestsPerMinute > 0 && cfg.Limits.MaxRequestsPerMinute < limitPerMinute {
		limitPerMinute = cfg.Limits.MaxRequestsPerMinute
	}
	tenantSent := w.sendTimesByTenant[tenant]
	tenantKept := tenantSent[:0]
	for _, t := range tenantSent {
		if t.After(cutoff) {
			tenantKept = append(tenantKept, t)
		}
	}
	if len(tenantKept) >= limitPerMinute {
		w.sendTimesByTenant[tenant] = tenantKept
		w.metricTenantLocked(tenant).RateLimited++
		w.mu.Unlock()
		return reject(ErrRateLimit)
	}
	if !tenantMode {
		w.sendTimes = append(w.sendTimes, now)
	}
	w.sendTimesByTenant[tenant] = append(tenantKept, now)
	w.costWindow = window
	call := &activeCall{
		cancel:      func() {},
		done:        make(chan struct{}),
		tenantID:    job.TenantID,
		workspaceID: job.WorkspaceID,
		generation:  job.Generation,
		policyRev:   job.PolicyRev,
		release:     release,
		tenant:      tenant,
		reserved:    worstCaseCost,
	}
	revokedCh := w.revokedCh
	activeKey := activeCallKey(tenantMode, job)
	w.active[activeKey] = call
	w.activeByTenant[tenant]++
	w.tenantReserved[tenant] = reserved + worstCaseCost
	w.mu.Unlock()
	var onRequestWritten func()
	if release != nil {
		onRequestWritten = onceRelease(release)
	}
	inv := Invocation{
		Job:                          job,
		BaseURL:                      cfg.BaseURL,
		Secret:                       secret,
		Model:                        profile.Model,
		TemplateID:                   tpl.ID,
		TemplateVersion:              tpl.Version,
		TemplateBody:                 tpl.Body,
		TemplateDigest:               tpl.Digest,
		MaxInputBytes:                profile.MaxInputBytes,
		MaxOutputTokens:              profile.MaxOutputTokens,
		MaxCostPerCallMicros:         maxCostPerCall,
		InputMicrosPerMillionTokens:  profile.InputMicrosPerMillionTokens,
		OutputMicrosPerMillionTokens: profile.OutputMicrosPerMillionTokens,
		OnRequestWritten:             onRequestWritten,
	}
	return inv, call, revokedCh, callScope{cfg: cfg, state: state, policyRev: policyRev, tenantMode: tenantMode}, nil
}

func activeCallKey(tenantMode bool, job Job) string {
	key := job.CallID
	if key == "" {
		key = job.AttemptID
	}
	if tenantMode {
		return tenantScopeKey(job.TenantID, job.WorkspaceID, job.Generation, job.PolicyRev) + "|" + key
	}
	return key
}

// Process executes one claimed job and finalizes its outbox row through the
// optional Acker. A failed acknowledgement leaves the row leased so expiry and
// redelivery remain the recovery path.
func (w *Worker) Process(ctx context.Context, job Job) error {
	err := w.process(ctx, job)
	if w != nil && w.acker != nil {
		_ = w.acker.Ack(ctx, job, err)
	}
	return err
}

// process executes one claimed job: pre-send revalidation, atomic attempt
// claim (pending->running), in-flight revocation/generation tracking, and
// pre-write-back revalidation. Any denial or revocation returns an error with
// zero invoker calls or zero write-backs.
func (w *Worker) process(ctx context.Context, job Job) error {
	if w == nil || w.invoker == nil {
		return ErrWorkerIncomplete
	}
	tenant := tenantKey(job.TenantID)
	w.recordQueueWait(job, w.now())
	w.recordDispatched(tenant)
	settled := false
	defer func() {
		if !settled {
			w.recordFailed(tenant)
		}
	}()
	if w.isRevoked() {
		return ErrRevoked
	}
	// Resolve invocation, then derive the cancellable call context and wire
	// the cancellation slot. resolveInvocation registers the slot atomically
	// before returning; attach the real cancel function here.
	inv, reg, revokedCh, scope, err := w.resolveInvocation(ctx, job)
	if err != nil {
		return err
	}
	tenantMode := w.tenantGate != nil
	key := activeCallKey(tenantMode, job)
	releaseFence := onceRelease(inv.OnRequestWritten)
	defer releaseFence()
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	window := time.Duration(scope.cfg.Limits.CostWindowMinutes) * time.Minute
	sent := false
	cleanup := func() {
		w.mu.Lock()
		if sent && reg.reserved > 0 {
			// The call may have reached the provider but its cost is unknown
			// (timeout, cancellation, transport error or missing usage). Keep
			// the full pre-call reservation as conservative spend until the
			// rolling window expires instead of releasing the budget.
			w.chargeReservationLocked(reg, w.now(), window)
		}
		w.releaseReservationLocked(reg)
		if w.active[key] == reg {
			w.removeActiveLocked(key, reg)
		}
		w.mu.Unlock()
	}
	defer cleanup()
	w.mu.Lock()
	if w.active[key] != reg {
		// Revoked and re-registered between resolve and attach.
		w.mu.Unlock()
		return ErrRevoked
	}
	reg.cancel = cancel
	w.mu.Unlock()

	// Claim the persisted attempt under its scope lock before any egress. The
	// store moves pending->running, persists the call id and releases the lock
	// before returning. A redelivered job finds the attempt already running or
	// terminal and is refused without calling the provider.
	if w.locker != nil {
		if err := w.locker.BeginCall(ctx, &job); err != nil {
			return err
		}
		// The claim may advance the optimistic attempt revision and capture
		// the authoritative attempt identity persisted under the scope lock.
		inv.Job = job
	}
	if w.isRevoked() || w.isScopeRevoked(job) {
		return ErrRevoked
	}

	var timer *time.Timer
	var timeoutCh <-chan time.Time
	if !job.Deadline.IsZero() {
		remaining := job.Deadline.Sub(w.now())
		if remaining <= 0 {
			return ErrDeadline
		}
		timer = time.NewTimer(remaining)
		defer timer.Stop()
		timeoutCh = timer.C
	}
	type outcome struct {
		result Result
		err    error
	}
	resultCh := make(chan outcome, 1)
	callStarted := w.now()
	sent = true
	go func() {
		res, ierr := w.invoker.Invoke(callCtx, inv)
		resultCh <- outcome{result: res, err: ierr}
	}()

	var result Result
	select {
	case <-revokedCh:
		cancel()
		w.cancelUnderlying(key, reg)
		return ErrRevoked
	case <-reg.done:
		cancel()
		w.cancelUnderlying(key, reg)
		return ErrRevoked
	case <-ctx.Done():
		cancel()
		w.cancelUnderlying(key, reg)
		return ctx.Err()
	case <-timeoutCh:
		cancel()
		w.cancelUnderlying(key, reg)
		return ErrDeadline
	case out := <-resultCh:
		if out.err != nil {
			return safeInvocationError(out.err)
		}
		result = out.result
	}
	if w.isRevoked() || w.isScopeRevoked(job) {
		return ErrRevoked
	}
	durationMS := w.now().Sub(callStarted).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}
	w.recordProviderResult(tenant, result, durationMS)
	if result.UsageKnown && result.CostMicros >= 0 {
		// Settle the reservation against actual observed usage. Unknown or
		// invalid usage leaves the reservation in place so cleanup
		// conservatively charges the pre-call upper bound.
		w.settleTenantReservation(reg, result.CostMicros, w.now(), window)
	}
	if result.CostMicros < 0 || (inv.MaxCostPerCallMicros > 0 && result.CostMicros > inv.MaxCostPerCallMicros) {
		w.recordCostLimitRejection()
		return ErrCostLimit
	}
	if result.ErrorCode == "" && !result.UsageKnown {
		// A billable success without provider usage cannot be costed; fail
		// closed instead of treating unknown cost as zero.
		return ErrCostUnknown
	}
	// Write-back rechecks the current generation/revocation, binding snapshot
	// and the pre-write-back guard. A stale in-flight result is dropped.
	if tenantMode {
		if providerAuthConfigFailure(result) {
			// A provider authentication or configuration failure marks this
			// tenant generation unavailable locally and in the shared primary
			// state before any write-back. Other instances, restarts and late
			// successful results therefore fail closed until an explicit
			// configuration change advances the generation.
			w.revokeTenantScope(job)
			markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			markErr := w.tenantGate.MarkGenerationUnavailable(markCtx, job)
			cancel()
			if markErr != nil {
				return ErrRevoked
			}
			return ErrRevoked
		}
		if err := w.writeBackTenant(ctx, job, result); err != nil {
			return err
		}
		settled = true
		if result.ErrorCode == "" {
			w.recordSucceeded(tenant)
		} else {
			w.recordFailed(tenant)
		}
		return nil
	}
	if _, err := w.checkSharedState(ctx, scope.cfg, job); err != nil {
		return err
	}
	if !job.Deadline.IsZero() && !w.now().Before(job.Deadline) {
		return ErrDeadline
	}
	if w.guard.AuthorizeWriteBack != nil {
		if err := w.guard.AuthorizeWriteBack(ctx, job); err != nil {
			return fmt.Errorf("%w: %v", ErrWriteBackDenied, err)
		}
	}
	// Last revocation check immediately before the transactional write.
	if w.isRevoked() {
		return ErrRevoked
	}
	if _, err := w.checkSharedState(ctx, scope.cfg, job); err != nil {
		return err
	}
	if w.writer == nil {
		return ErrWorkerIncomplete
	}
	if err := w.writer.WriteBack(ctx, job, result); err != nil {
		return fmt.Errorf("splitllm: external write-back failed: %w", err)
	}
	settled = true
	if result.ErrorCode == "" {
		w.recordSucceeded(tenant)
	} else {
		w.recordFailed(tenant)
	}
	return nil
}

// writeBackTenant performs the tenant-mode write-back under the shared tenant
// fence: it re-resolves the tenant scope from the primary database, rejects
// any generation, policy revision, disabled state or revoked-scope change,
// then commits the conditional write-back and only afterwards releases the
// fence so a concurrent tenant change can never interleave.
func (w *Worker) writeBackTenant(ctx context.Context, job Job, result Result) error {
	if w.isScopeRevoked(job) {
		return ErrRevoked
	}
	if !job.Deadline.IsZero() && !w.now().Before(job.Deadline) {
		return ErrDeadline
	}
	lease, err := w.tenantGate.LockWriteBack(ctx, job)
	if err != nil {
		if errors.Is(err, ErrRevoked) || errors.Is(err, ErrStale) {
			return ErrRevoked
		}
		return fmt.Errorf("%w: %v", ErrWriteBackDenied, err)
	}
	release := onceRelease(lease.Release)
	defer release()
	if err := checkTenantScope(lease.Scope, job); err != nil {
		return ErrRevoked
	}
	if !job.Deadline.IsZero() && !w.now().Before(job.Deadline) {
		return ErrDeadline
	}
	if w.guard.AuthorizeWriteBack != nil {
		if err := w.guard.AuthorizeWriteBack(ctx, job); err != nil {
			return fmt.Errorf("%w: %v", ErrWriteBackDenied, err)
		}
	}
	if w.writer == nil {
		return ErrWorkerIncomplete
	}
	if err := w.writer.WriteBack(ctx, job, result); err != nil {
		return fmt.Errorf("splitllm: external write-back failed: %w", err)
	}
	return nil
}

// releaseReservationLocked returns an in-flight pre-call budget reservation to
// the tenant's available budget. The caller must hold w.mu.
func (w *Worker) releaseReservationLocked(reg *activeCall) {
	if reg == nil || reg.reserved <= 0 {
		return
	}
	if reg.tenant != "" {
		remaining := w.tenantReserved[reg.tenant] - reg.reserved
		if remaining > 0 {
			w.tenantReserved[reg.tenant] = remaining
		} else {
			delete(w.tenantReserved, reg.tenant)
		}
	}
	reg.reserved = 0
}

// chargeReservationLocked converts an in-flight reservation into conservative
// spend for a call that may have been sent without a known actual cost. The
// upper bound stays in the rolling window until it expires. The caller must
// hold w.mu.
func (w *Worker) chargeReservationLocked(reg *activeCall, now time.Time, window time.Duration) {
	if reg == nil || reg.reserved <= 0 {
		return
	}
	amount := reg.reserved
	tenant := reg.tenant
	w.releaseReservationLocked(reg)
	w.addTenantSpendLocked(tenant, amount, now, window)
}

// settleTenantReservation releases the pre-call reservation and records the
// actual cost of a billable response. A known zero cost releases the full
// reservation without adding spend.
func (w *Worker) settleTenantReservation(reg *activeCall, actualMicros int64, now time.Time, window time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	tenant := reg.tenant
	w.releaseReservationLocked(reg)
	if actualMicros > 0 {
		w.addTenantSpendLocked(tenant, actualMicros, now, window)
	}
}

// removeActiveLocked frees an in-flight slot and its per-tenant concurrency
// accounting. The caller must hold w.mu.
func (w *Worker) removeActiveLocked(key string, reg *activeCall) {
	if call, ok := w.active[key]; !ok || call != reg {
		return
	}
	delete(w.active, key)
	if reg.tenant != "" {
		if remaining := w.activeByTenant[reg.tenant] - 1; remaining > 0 {
			w.activeByTenant[reg.tenant] = remaining
		} else {
			delete(w.activeByTenant, reg.tenant)
		}
	}
}

func (w *Worker) cancelUnderlying(key string, reg *activeCall) {
	w.mu.Lock()
	if call, ok := w.active[key]; ok && call == reg {
		call.cancelNow()
		w.removeActiveLocked(key, reg)
	}
	w.mu.Unlock()
}

func providerAuthConfigFailure(result Result) bool {
	switch result.ProviderStatus {
	case 401, 403, 404:
		return true
	default:
		return false
	}
}

// safeInvocationError maps an invoker failure to a fixed error classification
// without forwarding raw provider, transport or template text. Callers, logs,
// trackers and persisted job errors only observe safe sentinel errors.
func safeInvocationError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, ErrInvocationDeadline):
		return ErrDeadline
	case errors.Is(err, ErrInvocationRejected):
		return ErrInvocationRejected
	case errors.Is(err, ErrCredentialReflected):
		return ErrCredentialReflected
	case errors.Is(err, ErrSecretUnavailable):
		return ErrSecretUnavailable
	case errors.Is(err, ErrEgressDenied):
		return ErrEgressDenied
	case errors.Is(err, ErrEgressRedirect):
		return ErrEgressRedirect
	case errors.Is(err, ErrEgressTLS):
		return ErrEgressTLS
	case errors.Is(err, ErrResponseTooLarge):
		return ErrResponseTooLarge
	default:
		return ErrInvocationFailed
	}
}

// revokeTenantScope marks one tenant/workspace generation and policy revision
// unavailable in this worker and cancels the other in-flight calls bound to
// the same scope. Other tenants, workspaces and newer generations are
// unaffected.
func (w *Worker) revokeTenantScope(job Job) {
	w.mu.Lock()
	if w.revokedGenerations == nil {
		w.revokedGenerations = map[string]bool{}
	}
	w.revokedGenerations[tenantGenerationKey(job.TenantID, job.Generation)] = true
	for _, call := range w.active {
		if call == nil {
			continue
		}
		if call.tenantID == job.TenantID && call.generation == job.Generation {
			call.cancelNow()
		}
	}
	w.mu.Unlock()
}

// DispatchOnce refreshes state, claims at most one job and processes it.
func (w *Worker) DispatchOnce(ctx context.Context) (bool, error) {
	if w == nil || !w.Complete() {
		return false, ErrWorkerIncomplete
	}
	if err := w.RefreshState(ctx); err != nil {
		return false, err
	}
	job, err := w.source.Claim(ctx)
	if err != nil {
		return false, err
	}
	if job == nil {
		return false, nil
	}
	return true, w.Process(ctx, *job)
}

// Run polls the shared state and processes queued jobs until ctx is cancelled.
// State watching runs independently from the job-processing loop, so a disable
// or generation switch published by another instance cancels an in-flight call
// even while DispatchOnce is blocked waiting for the invoker. With no
// source/invoker/writer wired it still polls revocation state.
func (w *Worker) Run(ctx context.Context) {
	if w == nil {
		return
	}
	monitorTicker := time.NewTicker(w.pollInterval)
	defer monitorTicker.Stop()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		for {
			select {
			case <-ctx.Done():
				return
			case <-monitorTicker.C:
				_ = w.RefreshState(ctx)
			}
		}
	}()
	defer func() { <-monitorDone }()
	dispatchTicker := time.NewTicker(w.pollInterval)
	defer dispatchTicker.Stop()
	_ = w.RefreshState(ctx)
	for ctx.Err() == nil {
		if w.Complete() {
			for ctx.Err() == nil {
				dispatched, err := w.DispatchOnce(ctx)
				if err != nil || !dispatched {
					break
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-dispatchTicker.C:
		}
	}
}
