package splitllm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// SharedState is the multi-instance switch/generation row stored in
// collab.split_llm_config (name='current'). The digest is non-secret.
type SharedState struct {
	Enabled    bool
	Generation int64
	Digest     string
	Rev        int64
}

func (s SharedState) validate() error {
	if s.Rev < 1 {
		return errors.New("splitllm: shared state revision is invalid")
	}
	if s.Enabled {
		if s.Generation < 1 || strings.TrimSpace(s.Digest) == "" || len(s.Digest) > MaxDigestLength {
			return errors.New("splitllm: enabled shared state is incomplete")
		}
		return nil
	}
	if s.Generation < 0 || len(s.Digest) > MaxDigestLength {
		return errors.New("splitllm: disabled shared state is invalid")
	}
	return nil
}

// ChangeRecord is the non-secret audit record emitted for every publish. It
// carries the operator and change summary, never secret material.
type ChangeRecord struct {
	Operator      string
	ChangeSummary string
	Before        SharedState
	After         SharedState
	At            time.Time
}

// ChangeRecorder persists operator + change summary for configuration
// publication and rotation. Publish fails closed when it is not configured.
type ChangeRecorder interface {
	RecordSplitLLMConfigChange(ctx context.Context, rec ChangeRecord) error
}

// PublishRequest asks the shared state store to publish a configuration.
type PublishRequest struct {
	Operator      string
	ChangeSummary string
	Enabled       bool
	Generation    int64
	Digest        string
}

var (
	// ErrGenerationNotMonotonic reports an attempted generation regression or a
	// configuration change without a generation bump.
	ErrGenerationNotMonotonic = errors.New("splitllm: generation must increase for a configuration change")
	// ErrInvalidPublish reports malformed operator, summary or state fields.
	ErrInvalidPublish = errors.New("splitllm: invalid configuration publication")
	// ErrStateUnavailable reports a missing or unreadable shared state row.
	ErrStateUnavailable = errors.New("splitllm: shared state is unavailable")
)

// StateStore reads and atomically publishes the shared switch/generation row.
type StateStore interface {
	Load(ctx context.Context) (SharedState, error)
	Publish(ctx context.Context, req PublishRequest) (SharedState, error)
}

func validatePublishRequest(req PublishRequest) error {
	if strings.TrimSpace(req.Operator) == "" || len(req.Operator) > 128 {
		return ErrInvalidPublish
	}
	if strings.TrimSpace(req.ChangeSummary) == "" || len(req.ChangeSummary) > 1024 {
		return ErrInvalidPublish
	}
	if req.Generation < 0 || len(req.Digest) > MaxDigestLength {
		return ErrInvalidPublish
	}
	if req.Enabled && (req.Generation < 1 || strings.TrimSpace(req.Digest) == "") {
		return ErrInvalidPublish
	}
	return nil
}

// nextSharedState applies monotonic generation semantics to a publish.
func nextSharedState(cur SharedState, req PublishRequest) (SharedState, bool, error) {
	changed := req.Enabled != cur.Enabled || req.Digest != cur.Digest
	if req.Generation < cur.Generation {
		return SharedState{}, false, ErrGenerationNotMonotonic
	}
	if changed && req.Generation <= cur.Generation {
		// Disabling the switch may keep the current generation so in-flight
		// calls observe a stop flag without a generation bump. Enabling or any
		// other configuration change, including secret/template/model rotation,
		// requires a new generation.
		disablingOnly := !req.Enabled && cur.Enabled
		if !disablingOnly {
			return SharedState{}, false, ErrGenerationNotMonotonic
		}
	}
	if !changed && req.Generation == cur.Generation {
		return cur, false, nil
	}
	next := SharedState{
		Enabled:    req.Enabled,
		Generation: req.Generation,
		Digest:     req.Digest,
		Rev:        cur.Rev + 1,
	}
	if err := next.validate(); err != nil {
		return SharedState{}, false, ErrInvalidPublish
	}
	return next, true, nil
}

// PGQueryRower is the minimal query interface used by PGStateStore.
type PGQueryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PGBeginner starts the transaction that serializes publication.
type PGBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PGStateStore stores the shared state in collab.split_llm_config.
type PGStateStore struct {
	db       PGQueryRower
	tx       PGBeginner
	recorder ChangeRecorder
	now      func() time.Time
}

// NewPGStateStore builds the shared PostgreSQL state store. Publication
// requires recorder so the operator and change summary are always recorded.
func NewPGStateStore(db PGQueryRower, tx PGBeginner, recorder ChangeRecorder) *PGStateStore {
	if tx == nil {
		if beginner, ok := db.(PGBeginner); ok {
			tx = beginner
		}
	}
	return &PGStateStore{db: db, tx: tx, recorder: recorder, now: time.Now}
}

// Load reads the current shared row. A missing row fails closed.
func (s *PGStateStore) Load(ctx context.Context) (SharedState, error) {
	if s == nil || s.db == nil {
		return SharedState{}, ErrStateUnavailable
	}
	var state SharedState
	err := s.db.QueryRow(ctx, `
		SELECT enabled, generation, digest, rev
		FROM collab.split_llm_config
		WHERE name = 'current'
	`).Scan(&state.Enabled, &state.Generation, &state.Digest, &state.Rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return SharedState{}, ErrStateUnavailable
	}
	if err != nil {
		return SharedState{}, fmt.Errorf("splitllm: load shared state: %w", err)
	}
	if err := state.validate(); err != nil {
		return SharedState{}, ErrStateUnavailable
	}
	return state, nil
}

// Publish serializes publication with a row lock and enforces monotonic
// generations and mandatory operator/change-summary recording.
func (s *PGStateStore) Publish(ctx context.Context, req PublishRequest) (SharedState, error) {
	if s == nil || s.tx == nil || s.db == nil {
		return SharedState{}, ErrStateUnavailable
	}
	if s.recorder == nil {
		return SharedState{}, errors.New("splitllm: change recorder is required for publication")
	}
	if err := validatePublishRequest(req); err != nil {
		return SharedState{}, err
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return SharedState{}, fmt.Errorf("splitllm: begin publish transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var cur SharedState
	err = tx.QueryRow(ctx, `
		SELECT enabled, generation, digest, rev
		FROM collab.split_llm_config
		WHERE name = 'current'
		FOR UPDATE
	`).Scan(&cur.Enabled, &cur.Generation, &cur.Digest, &cur.Rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return SharedState{}, ErrStateUnavailable
	}
	if err != nil {
		return SharedState{}, fmt.Errorf("splitllm: lock shared state: %w", err)
	}
	if err := cur.validate(); err != nil {
		return SharedState{}, ErrStateUnavailable
	}
	next, changed, err := nextSharedState(cur, req)
	if err != nil {
		return SharedState{}, err
	}
	if !changed {
		if err := tx.Commit(ctx); err != nil {
			return SharedState{}, fmt.Errorf("splitllm: commit no-op publish: %w", err)
		}
		return cur, nil
	}
	var saved SharedState
	err = tx.QueryRow(ctx, `
		UPDATE collab.split_llm_config
		SET enabled = $1, generation = $2, digest = $3, rev = rev + 1, updated_at = now()
		WHERE name = 'current'
		RETURNING enabled, generation, digest, rev
	`, next.Enabled, next.Generation, next.Digest).Scan(&saved.Enabled, &saved.Generation, &saved.Digest, &saved.Rev)
	if err != nil {
		return SharedState{}, fmt.Errorf("splitllm: update shared state: %w", err)
	}
	record := ChangeRecord{
		Operator:      strings.TrimSpace(req.Operator),
		ChangeSummary: strings.TrimSpace(req.ChangeSummary),
		Before:        cur,
		After:         saved,
		At:            s.now().UTC(),
	}
	if err := s.recorder.RecordSplitLLMConfigChange(ctx, record); err != nil {
		return SharedState{}, fmt.Errorf("splitllm: record configuration change: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SharedState{}, fmt.Errorf("splitllm: commit publish transaction: %w", err)
	}
	return saved, nil
}

// MemoryStateStore is a concurrency-safe StateStore for tests.
type MemoryStateStore struct {
	mu       sync.RWMutex
	state    SharedState
	recorder ChangeRecorder
	now      func() time.Time
	changes  []ChangeRecord
}

// NewMemoryStateStore seeds a memory state store with an initial state.
func NewMemoryStateStore(initial SharedState, recorder ChangeRecorder) *MemoryStateStore {
	if initial.Rev < 1 {
		initial.Rev = 1
	}
	return &MemoryStateStore{state: initial, recorder: recorder, now: time.Now}
}

// Load returns the current memory state.
func (s *MemoryStateStore) Load(context.Context) (SharedState, error) {
	if s == nil {
		return SharedState{}, ErrStateUnavailable
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state, nil
}

// Publish applies the same monotonic and recording rules as PGStateStore.
func (s *MemoryStateStore) Publish(ctx context.Context, req PublishRequest) (SharedState, error) {
	if s == nil {
		return SharedState{}, ErrStateUnavailable
	}
	if s.recorder == nil {
		return SharedState{}, errors.New("splitllm: change recorder is required for publication")
	}
	if err := validatePublishRequest(req); err != nil {
		return SharedState{}, err
	}
	s.mu.Lock()
	cur := s.state
	next, changed, err := nextSharedState(cur, req)
	if err != nil {
		s.mu.Unlock()
		return SharedState{}, err
	}
	if !changed {
		s.mu.Unlock()
		return cur, nil
	}
	record := ChangeRecord{
		Operator:      strings.TrimSpace(req.Operator),
		ChangeSummary: strings.TrimSpace(req.ChangeSummary),
		Before:        cur,
		After:         next,
		At:            s.now().UTC(),
	}
	// Record before publishing so a recorder failure leaves the state intact.
	if err := s.recorder.RecordSplitLLMConfigChange(ctx, record); err != nil {
		s.mu.Unlock()
		return SharedState{}, fmt.Errorf("splitllm: record configuration change: %w", err)
	}
	s.state = next
	s.changes = append(s.changes, record)
	s.mu.Unlock()
	return next, nil
}

// Changes returns recorded change summaries for assertions.
func (s *MemoryStateStore) Changes() []ChangeRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]ChangeRecord{}, s.changes...)
}

// MemoryChangeRecorder captures publish records.
type MemoryChangeRecorder struct {
	mu      sync.Mutex
	records []ChangeRecord
}

func (r *MemoryChangeRecorder) RecordSplitLLMConfigChange(_ context.Context, rec ChangeRecord) error {
	r.mu.Lock()
	r.records = append(r.records, rec)
	r.mu.Unlock()
	return nil
}

func (r *MemoryChangeRecorder) Records() []ChangeRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ChangeRecord{}, r.records...)
}
