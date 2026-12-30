package collabv1

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"
)

// SplitReceipt is the persisted idempotency receipt of a split write.
type SplitReceipt struct {
	TenantID    string
	ActorID     string
	Operation   string
	Key         string
	RequestHash string
	BatchID     string
	StatusCode  int
	Response    json.RawMessage
	CreatedAt   time.Time
}

// SplitProgressRecord is the derived read-only research status of one object.
type SplitProgressRecord struct {
	TenantID    string
	Kind        string
	ID          string
	BaselineID  string
	Value       string
	SourceEvent string
	PolicyRev   int64
	UpdatedAt   time.Time
}

// SplitSyncEvent is one recorded status mapping/sync event.
type SplitSyncEvent struct {
	ID         string
	TenantID   string
	EventKey   string
	CausalID   string
	TargetKind string
	TargetID   string
	BaselineID string
	FromValue  string
	ToValue    string
	Rule       string
	ActorID    string
	CreatedAt  time.Time
	Status     string
	ErrorCode  string
}

// SplitPolicyStore persists per-template split policies.
type SplitPolicyStore interface {
	GetPolicy(ctx context.Context, templateID string) (int64, SplitPolicyConfig, *Error)
	PutPolicy(ctx context.Context, templateID string, expectedRev int64, cfg SplitPolicyConfig, actor string, now time.Time) (int64, SplitPolicyConfig, *Error)
}

// SplitStore persists batches and their supporting records.
type SplitStore interface {
	SplitPolicyStore
	CreateBatch(ctx context.Context, b SplitBatch) *Error
	GetBatch(ctx context.Context, tenantID, id string) (SplitBatch, *Error)
	SaveBatch(ctx context.Context, b SplitBatch, expectedRev int64) *Error
	AddAttempt(ctx context.Context, a SplitAttempt) *Error
	UpdateAttempt(ctx context.Context, a SplitAttempt) *Error
	AddOrigin(ctx context.Context, o SplitOrigin) *Error
	FindOrigin(ctx context.Context, tenantID, parentKind, parentID, baselineID, kind, fingerprint string) (SplitOrigin, bool, *Error)
	ListOriginsByBatch(ctx context.Context, tenantID, batchID string) ([]SplitOrigin, *Error)
	GetReceipt(ctx context.Context, tenantID, actorID, operation, key string) (SplitReceipt, bool, *Error)
	PutReceipt(ctx context.Context, r SplitReceipt) *Error
	GetProgress(ctx context.Context, tenantID, kind, id, baselineID string) (SplitProgressRecord, bool, *Error)
	ListProgress(ctx context.Context, tenantID, kind, id string) ([]SplitProgressRecord, *Error)
	PutProgress(ctx context.Context, p SplitProgressRecord) *Error
	RecordSyncEvent(ctx context.Context, ev SplitSyncEvent) (bool, *Error)
	ListSyncEvents(ctx context.Context, tenantID string, limit int) ([]SplitSyncEvent, *Error)
	GetSyncEvent(ctx context.Context, tenantID, id string) (SplitSyncEvent, bool, *Error)
	UpdateSyncEvent(ctx context.Context, ev SplitSyncEvent) *Error
}

// MemorySplitStore is a concurrency-safe in-memory SplitStore for tests and
// non-durable local runs.
type MemorySplitStore struct {
	mu       sync.Mutex
	batches  map[string]SplitBatch
	policies map[string]memorySplitPolicy
	receipts map[string]SplitReceipt
	origins  map[string]SplitOrigin
	progress map[string]SplitProgressRecord
	events   map[string]SplitSyncEvent
	syncMu   sync.Mutex
}

type memorySplitPolicy struct {
	rev    int64
	config SplitPolicyConfig
}

// NewMemorySplitStore constructs an empty memory split store.
func NewMemorySplitStore() *MemorySplitStore {
	return &MemorySplitStore{
		batches:  map[string]SplitBatch{},
		policies: map[string]memorySplitPolicy{},
		receipts: map[string]SplitReceipt{},
		origins:  map[string]SplitOrigin{},
		progress: map[string]SplitProgressRecord{},
		events:   map[string]SplitSyncEvent{},
	}
}

func splitCloneBatch(b SplitBatch) SplitBatch {
	out := b
	out.Scope = b.Scope
	out.Steps = append([]SplitStep(nil), b.Steps...)
	out.Nodes = append([]SplitNode(nil), b.Nodes...)
	out.Attempts = append([]SplitAttempt(nil), b.Attempts...)
	out.Result = append([]SplitResultItem(nil), b.Result...)
	out.Snapshot = cloneSplitSnapshot(b.Snapshot)
	return out
}

func cloneSplitSnapshot(s SplitSnapshot) SplitSnapshot {
	out := s
	out.Ancestors = make(map[string]string, len(s.Ancestors))
	for k, v := range s.Ancestors {
		out.Ancestors[k] = v
	}
	out.SolutionRefs = append([]string(nil), s.SolutionRefs...)
	return out
}

func splitBatchKey(tenantID, id string) string { return tenantID + "|" + id }

func (m *MemorySplitStore) GetPolicy(_ context.Context, templateID string) (int64, SplitPolicyConfig, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.policies[templateID]
	if !ok {
		return 0, DefaultSplitPolicy(), nil
	}
	return p.rev, cloneSplitPolicy(p.config), nil
}

func (m *MemorySplitStore) PutPolicy(_ context.Context, templateID string, expectedRev int64, cfg SplitPolicyConfig, _ string, _ time.Time) (int64, SplitPolicyConfig, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.policies[templateID]
	if expectedRev >= 0 && expectedRev != cur.rev {
		return cur.rev, cloneSplitPolicy(cur.config), ErrRevConflict("split policy rev changed")
	}
	rev := cur.rev + 1
	m.policies[templateID] = memorySplitPolicy{rev: rev, config: cloneSplitPolicy(cfg)}
	return rev, cloneSplitPolicy(cfg), nil
}

func (m *MemorySplitStore) CreateBatch(_ context.Context, b SplitBatch) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := splitBatchKey(b.TenantID, b.ID)
	if _, exists := m.batches[key]; exists {
		return ErrRevConflict("batch already exists")
	}
	m.batches[key] = splitCloneBatch(b)
	return nil
}

func (m *MemorySplitStore) GetBatch(_ context.Context, tenantID, id string) (SplitBatch, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.batches[splitBatchKey(tenantID, id)]
	if !ok {
		return SplitBatch{}, ErrNotFound()
	}
	return splitCloneBatch(b), nil
}

func (m *MemorySplitStore) SaveBatch(_ context.Context, b SplitBatch, expectedRev int64) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := splitBatchKey(b.TenantID, b.ID)
	cur, ok := m.batches[key]
	if !ok {
		return ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ErrRevConflict("batch rev changed")
	}
	out := splitCloneBatch(b)
	if out.Rev <= cur.Rev {
		out.Rev = cur.Rev + 1
	}
	m.batches[key] = out
	return nil
}

func (m *MemorySplitStore) AddAttempt(_ context.Context, a SplitAttempt) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := splitBatchKey(a.TenantID, a.BatchID)
	b, ok := m.batches[key]
	if !ok {
		return ErrNotFound()
	}
	b.Attempts = append(b.Attempts, a)
	m.batches[key] = b
	return nil
}

func (m *MemorySplitStore) UpdateAttempt(_ context.Context, a SplitAttempt) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := splitBatchKey(a.TenantID, a.BatchID)
	b, ok := m.batches[key]
	if !ok {
		return ErrNotFound()
	}
	for i := range b.Attempts {
		if b.Attempts[i].Step == a.Step && b.Attempts[i].Attempt == a.Attempt {
			b.Attempts[i] = a
			m.batches[key] = b
			return nil
		}
	}
	return ErrNotFound()
}

func splitOriginKey(tenantID, parentKind, parentID, baselineID, kind, fingerprint string) string {
	return tenantID + "|" + parentKind + "|" + parentID + "|" + baselineID + "|" + kind + "|" + fingerprint
}

func (m *MemorySplitStore) AddOrigin(_ context.Context, o SplitOrigin) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := splitOriginKey(o.TenantID, o.ParentKind, o.ParentID, o.BaselineID, o.Kind, o.Fingerprint)
	if _, exists := m.origins[key]; exists {
		return ErrRevConflict("origin already exists")
	}
	m.origins[key] = o
	return nil
}

func (m *MemorySplitStore) FindOrigin(_ context.Context, tenantID, parentKind, parentID, baselineID, kind, fingerprint string) (SplitOrigin, bool, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.origins[splitOriginKey(tenantID, parentKind, parentID, baselineID, kind, fingerprint)]
	return o, ok, nil
}

func (m *MemorySplitStore) ListOriginsByBatch(_ context.Context, tenantID, batchID string) ([]SplitOrigin, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SplitOrigin{}
	for _, o := range m.origins {
		if o.TenantID == tenantID && o.BatchID == batchID {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LocalID < out[j].LocalID })
	return out, nil
}

func splitReceiptKey(tenantID, actorID, operation, key string) string {
	return tenantID + "|" + actorID + "|" + operation + "|" + key
}

func (m *MemorySplitStore) GetReceipt(_ context.Context, tenantID, actorID, operation, key string) (SplitReceipt, bool, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.receipts[splitReceiptKey(tenantID, actorID, operation, key)]
	return r, ok, nil
}

func (m *MemorySplitStore) PutReceipt(_ context.Context, r SplitReceipt) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.receipts[splitReceiptKey(r.TenantID, r.ActorID, r.Operation, r.Key)] = r
	return nil
}

func splitProgressKey(tenantID, kind, id, baselineID string) string {
	return tenantID + "|" + kind + "|" + id + "|" + baselineID
}

func (m *MemorySplitStore) GetProgress(_ context.Context, tenantID, kind, id, baselineID string) (SplitProgressRecord, bool, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.progress[splitProgressKey(tenantID, kind, id, baselineID)]
	return p, ok, nil
}

func (m *MemorySplitStore) ListProgress(_ context.Context, tenantID, kind, id string) ([]SplitProgressRecord, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SplitProgressRecord{}
	for _, p := range m.progress {
		if p.TenantID == tenantID && p.Kind == kind && p.ID == id {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BaselineID < out[j].BaselineID })
	return out, nil
}

func (m *MemorySplitStore) PutProgress(_ context.Context, p SplitProgressRecord) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.progress[splitProgressKey(p.TenantID, p.Kind, p.ID, p.BaselineID)] = p
	return nil
}

func (m *MemorySplitStore) RecordSyncEvent(_ context.Context, ev SplitSyncEvent) (bool, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ev.TenantID + "|" + ev.EventKey + "|" + ev.TargetKind + "|" + ev.TargetID
	for _, existing := range m.events {
		if existing.TenantID == ev.TenantID && existing.EventKey == ev.EventKey &&
			existing.TargetKind == ev.TargetKind && existing.TargetID == ev.TargetID {
			return false, nil
		}
	}
	_ = key
	m.events[ev.ID] = ev
	return true, nil
}

func (m *MemorySplitStore) ListSyncEvents(_ context.Context, tenantID string, limit int) ([]SplitSyncEvent, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SplitSyncEvent{}
	for _, ev := range m.events {
		if ev.TenantID == tenantID {
			out = append(out, ev)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemorySplitStore) GetSyncEvent(_ context.Context, tenantID, id string) (SplitSyncEvent, bool, *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev, ok := m.events[id]
	if !ok || ev.TenantID != tenantID {
		return SplitSyncEvent{}, false, nil
	}
	return ev, true, nil
}

func (m *MemorySplitStore) UpdateSyncEvent(_ context.Context, ev SplitSyncEvent) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.events[ev.ID]; !ok {
		return ErrNotFound()
	}
	m.events[ev.ID] = ev
	return nil
}
