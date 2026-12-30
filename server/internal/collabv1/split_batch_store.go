package collabv1

import (
	"context"
	"sort"
	"sync"
)

// SplitSourceLocker row-locks the split source chain inside the active commit
// transaction in the documented lock order (batch, requirement, baseline,
// template, epic, solution, story, issue). PostgreSQL implementations lock
// rows FOR UPDATE; the no-op implementation leaves memory-backed tests
// unaffected.
type SplitSourceLocker interface {
	LockSplitSource(ctx context.Context, tenantID, kind, sourceID, baselineID string) *Error
}

// NopSplitSourceLocker performs no row locking.
type NopSplitSourceLocker struct{}

func (NopSplitSourceLocker) LockSplitSource(context.Context, string, string, string, string) *Error {
	return nil
}

// SplitTargetWriteRequest is the input handed to a per-layer transactional
// write port when a confirmed node is created.
type SplitTargetWriteRequest struct {
	Identity          Identity
	BatchID           string
	Scope             Scope
	SourceKind        string
	SourceID          string
	SourceRev         int64
	TemplateID        string
	TemplateRev       int64
	PolicyRev         int64
	BaselineID        string
	ExistingPrimaryID string
	// TemplateRequiresSolution mirrors the source template rule evaluated by
	// the resolver so writers can enforce the solution gate inside the commit
	// transaction even when the parent epic was created earlier in the batch.
	TemplateRequiresSolution bool
	// TemplateFields carries the pinned trusted template's custom field
	// definitions so target writers validate node custom values by definition
	// and type inside the confirmation transaction.
	TemplateFields []FieldDef
	Node           SplitNode
	Depth          int
	Origin         string
	AttemptID      string
	Edited         bool
	Reason         string
	// Parent is nil for a root node (the parent is the split source). For an
	// existing-primary sub_issue append root it names the locked primary issue.
	Parent *SplitCreatedTarget
}

// SplitCreatedTarget identifies a target object created or reused at commit.
type SplitCreatedTarget struct {
	LocalID string
	Kind    string
	ID      string
	Code    string
}

// SplitTargetWriteResult is returned by a write port after creating one node.
type SplitTargetWriteResult struct {
	ID   string
	Code string
}

// SplitTargetWriter creates one target object inside the active commit
// transaction. PostgreSQL-wired writers receive ctx carrying the transaction
// (use bindTxDB-backed stores) and must not commit or publish; rollback is
// owned by the framework. Test ports record created objects through
// tx.RecordTarget so rollback discards them with the rest of the transaction.
type SplitTargetWriter interface {
	CreateSplitTarget(ctx context.Context, tx SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error)
}

// SplitGenerationRequest describes the first agent layer of a batch. Later
// slices plug a layered scheduler behind SplitGenerationPort.
type SplitGenerationRequest struct {
	Identity     Identity
	BatchID      string
	Scope        Scope
	Step         string
	Attempt      int
	AgentID      string
	TreeHash     string
	SnapshotHash string
}

// SplitGenerationStart identifies the task/run row created for a started
// generation attempt so attempts and confirmation audit can reference it.
type SplitGenerationStart struct {
	TaskID string
	RunID  string
}

// SplitGenerationPort starts or retries an agent candidate generation layer.
// A nil port disables agent layers with PORT_UNAVAILABLE.
type SplitGenerationPort interface {
	StartSplitGeneration(ctx context.Context, req SplitGenerationRequest) (SplitGenerationStart, *Error)
}

// Split fault injection phases. Tests and drills use these to simulate
// failures around the confirmation transaction boundaries.
const (
	SplitFaultConfirmAfterLock    = "confirm.after_lock"
	SplitFaultConfirmWriteNode    = "confirm.write_node"
	SplitFaultConfirmAfterNode    = "confirm.after_node"
	SplitFaultConfirmBeforeCommit = "confirm.before_commit"
	SplitFaultCreateAfterBatch    = "create.after_batch"
	SplitFaultTreeAfterUpdate     = "tree.after_update"
)

// SplitFaultPoint identifies one confirmation transaction point.
type SplitFaultPoint struct {
	Phase   string
	BatchID string
	LocalID string
	Kind    string
	Index   int
}

// SplitFaultInjector is the fault-injection port for split transactions. It
// returns nil to continue or an *Error to abort the current transaction.
type SplitFaultInjector interface {
	TripSplitFault(ctx context.Context, point SplitFaultPoint) *Error
}

// MemorySplitFaultInjector injects one configured failure phase and optional
// node local id. It is concurrency-safe and used by unit and integration
// tests of rollback behavior.
type MemorySplitFaultInjector struct {
	mu    sync.Mutex
	point SplitFaultPoint
	err   *Error
}

// FailSplitAt configures the next matching fault point.
func (f *MemorySplitFaultInjector) FailSplitAt(point SplitFaultPoint, err *Error) {
	if f == nil {
		return
	}
	if err == nil {
		err = newError(503, "FAULT_INJECTED", "injected split fault at "+point.Phase, point.Kind)
	}
	f.mu.Lock()
	f.point = point
	f.err = err
	f.mu.Unlock()
}

// Clear removes the configured fault.
func (f *MemorySplitFaultInjector) Clear() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.point = SplitFaultPoint{}
	f.err = nil
	f.mu.Unlock()
}

func (f *MemorySplitFaultInjector) TripSplitFault(_ context.Context, point SplitFaultPoint) *Error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err == nil {
		return nil
	}
	if f.point.Phase != point.Phase {
		return nil
	}
	if f.point.LocalID != "" && f.point.LocalID != point.LocalID {
		return nil
	}
	if f.point.Kind != "" && f.point.Kind != point.Kind {
		return nil
	}
	return f.err
}

// SplitTx is the active split transaction handed to the confirmation engine
// and write ports.
type SplitTx interface {
	LockBatch(ctx context.Context, tenantID, batchID string) (SplitBatchRecord, *Error)
	FindReceipt(ctx context.Context, scope Scope, actor, operation, key string) (SplitReceiptRecord, bool, *Error)
	PutReceipt(ctx context.Context, rec SplitReceiptRecord) *Error
	CreateBatch(ctx context.Context, rec SplitBatchRecord) *Error
	UpdateBatch(ctx context.Context, rec SplitBatchRecord) *Error
	AddOrigin(ctx context.Context, rec SplitOriginRecord) *Error
	FindOrigin(ctx context.Context, scope Scope, parentKind, parentID, baselineID, kind, fingerprint string) (SplitOriginRecord, bool, *Error)
	RecordTarget(ctx context.Context, rec SplitRecordedTarget) *Error
	RecordConfirmationEvent(ctx context.Context, ev SplitConfirmationEvent) *Error
}

// SplitBatchStore persists batches, receipts, origins and confirmation events.
type SplitBatchStore interface {
	GetBatch(ctx context.Context, tenantID, batchID string) (SplitBatchRecord, *Error)
	GetReceipt(ctx context.Context, scope Scope, actor, operation, key string) (SplitReceiptRecord, bool, *Error)
	RunSplitTx(ctx context.Context, scope Scope, lockKeys []string, fn func(ctx context.Context, tx SplitTx) *Error) *Error
}

// SplitOriginQuery filters split_origin rows for reverse lookups. Scope is
// required and restricts results to one tenant and scope; the other empty
// fields match any value.
type SplitOriginQuery struct {
	Scope      Scope
	ParentKind string
	ParentID   string
	BaselineID string
	Kind       string
	TargetID   string
	BatchID    string
	Limit      int
}

const (
	splitOriginDefaultLimit = 50
	splitOriginMaxLimit     = 500
)

// validateSplitOriginQuery enforces the same contract for memory and
// PostgreSQL stores: an exact valid scope is mandatory and optional UUID/text
// filters must be well formed.
func validateSplitOriginQuery(query SplitOriginQuery) *Error {
	if err := query.Scope.Validate(); err != nil {
		return err
	}
	if len(query.ParentKind) > 64 {
		return ErrInvalidField("parent_kind", "parent_kind is too long")
	}
	if len(query.Kind) > 64 {
		return ErrInvalidField("kind", "kind is too long")
	}
	for _, check := range []struct {
		field string
		value string
	}{
		{"parent_id", query.ParentID},
		{"baseline_id", query.BaselineID},
		{"target_id", query.TargetID},
		{"batch_id", query.BatchID},
	} {
		if check.value != "" && !ValidUUID(check.value) {
			return ErrInvalidField(check.field, check.field+" must be a UUID")
		}
	}
	return nil
}

func splitOriginQueryLimit(limit int) int {
	if limit <= 0 {
		return splitOriginDefaultLimit
	}
	if limit > splitOriginMaxLimit {
		return splitOriginMaxLimit
	}
	return limit
}

// SplitOriginReader is implemented by batch stores that support reverse
// lookups of committed split origins by source parent or created target.
type SplitOriginReader interface {
	ListOrigins(ctx context.Context, query SplitOriginQuery) ([]SplitOriginRecord, *Error)
}

type splitMemoryState struct {
	batches  map[string]SplitBatchRecord
	receipts map[string]SplitReceiptRecord
	origins  map[string]SplitOriginRecord
	targets  []SplitRecordedTarget
	events   []SplitConfirmationEvent
}

func newSplitMemoryState() *splitMemoryState {
	return &splitMemoryState{
		batches:  map[string]SplitBatchRecord{},
		receipts: map[string]SplitReceiptRecord{},
		origins:  map[string]SplitOriginRecord{},
	}
}

func (s *splitMemoryState) clone() *splitMemoryState {
	out := newSplitMemoryState()
	for k, v := range s.batches {
		out.batches[k] = cloneSplitBatchRecord(v)
	}
	for k, v := range s.receipts {
		copied := v
		copied.Response = append([]byte{}, v.Response...)
		out.receipts[k] = copied
	}
	for k, v := range s.origins {
		out.origins[k] = v
	}
	out.targets = append([]SplitRecordedTarget{}, s.targets...)
	out.events = append([]SplitConfirmationEvent{}, s.events...)
	return out
}

// MemorySplitStore is a concurrency-safe in-memory SplitBatchStore. Its
// transaction serializes globally, clones state and swaps on commit so any
// returned error (including a last-node write failure) rolls back every split
// row, receipt, origin, target journal entry and event atomically.
type MemorySplitStore struct {
	mu    sync.Mutex
	state *splitMemoryState
}

func NewMemorySplitStore() *MemorySplitStore {
	return &MemorySplitStore{state: newSplitMemoryState()}
}

func memoryBatchKey(tenantID, batchID string) string { return tenantID + "|" + batchID }

func memoryReceiptKey(scope Scope, actor, operation, key string) string {
	return scope.TenantID + "|" + string(scope.Kind) + "|" + scope.ScopeKey() + "|" + actor + "|" + operation + "|" + key
}

func memoryOriginKey(scope Scope, parentKind, parentID, baselineID, kind, fingerprint string) string {
	return scope.TenantID + "|" + string(scope.Kind) + "|" + scope.ScopeKey() + "|" + parentKind + "|" + parentID + "|" + baselineID + "|" + kind + "|" + fingerprint
}

func (m *MemorySplitStore) GetBatch(_ context.Context, tenantID, batchID string) (SplitBatchRecord, *Error) {
	if m == nil {
		return SplitBatchRecord{}, ErrInternal()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.state.batches[memoryBatchKey(tenantID, batchID)]
	if !ok {
		return SplitBatchRecord{}, ErrNotFound()
	}
	return cloneSplitBatchRecord(rec), nil
}

func (m *MemorySplitStore) GetReceipt(_ context.Context, scope Scope, actor, operation, key string) (SplitReceiptRecord, bool, *Error) {
	if m == nil {
		return SplitReceiptRecord{}, false, ErrInternal()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.state.receipts[memoryReceiptKey(scope, actor, operation, key)]
	if !ok {
		return SplitReceiptRecord{}, false, nil
	}
	copied := rec
	copied.Response = append([]byte{}, rec.Response...)
	return copied, true, nil
}

func (m *MemorySplitStore) RunSplitTx(ctx context.Context, _ Scope, _ []string, fn func(ctx context.Context, tx SplitTx) *Error) *Error {
	if m == nil {
		return ErrInternal()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	working := m.state.clone()
	tx := &memorySplitTx{state: working}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	m.state = working
	return nil
}

// Targets returns the committed target journal entries.
func (m *MemorySplitStore) Targets() []SplitRecordedTarget {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]SplitRecordedTarget{}, m.state.targets...)
}

// Events returns the committed confirmation events.
func (m *MemorySplitStore) Events() []SplitConfirmationEvent {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]SplitConfirmationEvent{}, m.state.events...)
}

// ListOrigins returns committed origin rows matching the reverse-lookup query.
func (m *MemorySplitStore) ListOrigins(_ context.Context, query SplitOriginQuery) ([]SplitOriginRecord, *Error) {
	if m == nil {
		return nil, ErrInternal()
	}
	if err := validateSplitOriginQuery(query); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SplitOriginRecord, 0)
	for _, rec := range m.state.origins {
		if rec.Scope.TenantID != query.Scope.TenantID {
			continue
		}
		if rec.Scope.Kind != query.Scope.Kind || rec.Scope.ScopeKey() != query.Scope.ScopeKey() {
			continue
		}
		if query.ParentKind != "" && rec.ParentKind != query.ParentKind {
			continue
		}
		if query.ParentID != "" && rec.ParentID != query.ParentID {
			continue
		}
		if query.BaselineID != "" && rec.BaselineID != query.BaselineID {
			continue
		}
		if query.Kind != "" && rec.Kind != query.Kind {
			continue
		}
		if query.TargetID != "" && rec.TargetID != query.TargetID {
			continue
		}
		if query.BatchID != "" && rec.BatchID != query.BatchID {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].BatchID != out[j].BatchID {
			return out[i].BatchID < out[j].BatchID
		}
		return out[i].LocalID < out[j].LocalID
	})
	limit := splitOriginQueryLimit(query.Limit)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Origins returns the committed origin records.
func (m *MemorySplitStore) Origins() []SplitOriginRecord {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SplitOriginRecord, 0, len(m.state.origins))
	for _, rec := range m.state.origins {
		out = append(out, rec)
	}
	return out
}

type memorySplitTx struct {
	state *splitMemoryState
}

func (t *memorySplitTx) LockBatch(_ context.Context, tenantID, batchID string) (SplitBatchRecord, *Error) {
	rec, ok := t.state.batches[memoryBatchKey(tenantID, batchID)]
	if !ok {
		return SplitBatchRecord{}, ErrNotFound()
	}
	return cloneSplitBatchRecord(rec), nil
}

func (t *memorySplitTx) FindReceipt(_ context.Context, scope Scope, actor, operation, key string) (SplitReceiptRecord, bool, *Error) {
	rec, ok := t.state.receipts[memoryReceiptKey(scope, actor, operation, key)]
	if !ok {
		return SplitReceiptRecord{}, false, nil
	}
	copied := rec
	copied.Response = append([]byte{}, rec.Response...)
	return copied, true, nil
}

func (t *memorySplitTx) PutReceipt(_ context.Context, rec SplitReceiptRecord) *Error {
	key := memoryReceiptKey(rec.Scope, rec.Actor, rec.Operation, rec.Key)
	if _, exists := t.state.receipts[key]; exists {
		return ErrInternal()
	}
	copied := rec
	copied.Response = append([]byte{}, rec.Response...)
	t.state.receipts[key] = copied
	return nil
}

func (t *memorySplitTx) CreateBatch(_ context.Context, rec SplitBatchRecord) *Error {
	key := memoryBatchKey(rec.Scope.TenantID, rec.ID)
	if _, exists := t.state.batches[key]; exists {
		return ErrRevConflict("batch already exists")
	}
	t.state.batches[key] = cloneSplitBatchRecord(rec)
	return nil
}

func (t *memorySplitTx) UpdateBatch(_ context.Context, rec SplitBatchRecord) *Error {
	key := memoryBatchKey(rec.Scope.TenantID, rec.ID)
	cur, ok := t.state.batches[key]
	if !ok {
		return ErrNotFound()
	}
	if cur.Rev+1 != rec.Rev {
		return ErrRevConflict("")
	}
	t.state.batches[key] = cloneSplitBatchRecord(rec)
	return nil
}

func (t *memorySplitTx) AddOrigin(_ context.Context, rec SplitOriginRecord) *Error {
	key := memoryOriginKey(rec.Scope, rec.ParentKind, rec.ParentID, rec.BaselineID, rec.Kind, rec.Fingerprint)
	if _, exists := t.state.origins[key]; exists {
		return newError(409, "ALREADY_LINKED", "an identical object already exists: "+rec.TargetID, "nodes["+rec.LocalID+"]")
	}
	t.state.origins[key] = rec
	return nil
}

func (t *memorySplitTx) FindOrigin(_ context.Context, scope Scope, parentKind, parentID, baselineID, kind, fingerprint string) (SplitOriginRecord, bool, *Error) {
	rec, ok := t.state.origins[memoryOriginKey(scope, parentKind, parentID, baselineID, kind, fingerprint)]
	return rec, ok, nil
}

func (t *memorySplitTx) RecordTarget(_ context.Context, rec SplitRecordedTarget) *Error {
	t.state.targets = append(t.state.targets, rec)
	return nil
}

func (t *memorySplitTx) RecordConfirmationEvent(_ context.Context, ev SplitConfirmationEvent) *Error {
	t.state.events = append(t.state.events, ev)
	return nil
}

var (
	_ SplitBatchStore = (*MemorySplitStore)(nil)
	_ SplitTx         = (*memorySplitTx)(nil)
)
